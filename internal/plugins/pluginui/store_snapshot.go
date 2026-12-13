package pluginui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"block/internal/fuzzy"
	"block/internal/plugins"
)

// The App Store renders every frame, but its inputs (catalog, installed set,
// query, filters) change rarely. Source detection for installed plugins reads
// provenance files from disk, so the derived listing is cached in two layers:
// a base layer keyed by catalog + installed set, and a view layer keyed by the
// user's query, source filter and sort order.

type storeBaseItem struct {
	entry       plugins.StoreAppEntry
	installed   plugins.InstalledApp
	isInstalled bool
	source      string
	downloads   int
}

type storeBaseSnapshot struct {
	key       string
	items     []storeBaseItem
	updatable []plugins.StoreAppEntry
}

type storeViewSnapshot struct {
	key       string
	cards     []storeCard
	catCounts map[plugins.Category]int
}

func storeBaseKey(catalog *plugins.StoreIndex, installed []plugins.InstalledApp) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%p|", catalog)
	for _, app := range installed {
		b.WriteString(app.Manifest.ID)
		b.WriteByte('@')
		b.WriteString(app.Manifest.Version)
		b.WriteByte('@')
		b.WriteString(app.InstallDir)
		if app.NeedsUpdate {
			b.WriteByte('!')
		}
		if app.Dev {
			b.WriteByte('D')
		}
		b.WriteByte(';')
	}
	return b.String()
}

func (c *Controller) storeBase() *storeBaseSnapshot {
	if c == nil || c.sup == nil {
		return &storeBaseSnapshot{}
	}
	catalog := c.sup.Catalog()
	installed := c.sup.Installed()
	key := storeBaseKey(catalog, installed)
	if c.storeBaseSnap != nil && c.storeBaseSnap.key == key {
		return c.storeBaseSnap
	}
	installedMap := make(map[string]plugins.InstalledApp, len(installed))
	for _, app := range installed {
		installedMap[app.Manifest.ID] = app
	}
	entries := buildStoreEntries(catalog, installed)
	snap := &storeBaseSnapshot{key: key, items: make([]storeBaseItem, 0, len(entries))}
	for _, entry := range entries {
		app, isInstalled := installedMap[entry.ID]
		snap.items = append(snap.items, storeBaseItem{
			entry:       entry,
			installed:   app,
			isInstalled: isInstalled,
			source:      storeAppSource(c, entry, app, isInstalled),
			downloads:   max(0, entry.Downloads),
		})
		if isInstalled && entry.ID != plugins.DiagnosticsPluginID && storeEntryHasUpdate(entry, app) {
			snap.updatable = append(snap.updatable, entry)
		}
	}
	c.storeBaseSnap = snap
	c.storeViewSnap = nil
	return snap
}

// storeView keeps search relevance first, then uses the chosen catalogue order.
// New arrivals use the first successful listing, never the latest release date.
func (c *Controller) storeView(locale string) *storeViewSnapshot {
	base := c.storeBase()
	query := strings.TrimSpace(c.storeQuery)
	key := base.key + "\x00" + locale + "\x00" + query + "\x00" + c.storeSource + "\x00" + c.storeSort
	if c.storeViewSnap != nil && c.storeViewSnap.key == key {
		return c.storeViewSnap
	}
	type scored struct {
		card  storeCard
		score int
		name  string
		date  time.Time
	}
	list := make([]scored, 0, len(base.items))
	for _, it := range base.items {
		entry := it.entry
		// Vellum already has its own Settings entry on these platforms.
		// Keep it searchable, and expose updates and reinstalls normally.
		if query == "" && plugins.IsDefaultShell(entry.ID) && it.isInstalled && !storeEntryHasUpdate(entry, it.installed) {
			continue
		}
		if c.storeSource != "" && c.storeSource != it.source {
			continue
		}
		// Code highlighting packs stay out of the browsing list; they only
		// surface when searched for or already installed.
		if query == "" && !it.isInstalled && entry.EffectiveCategory() == plugins.CategoryLanguage {
			continue
		}
		score := 0
		if query != "" {
			primary := []string{
				entry.Name.Resolve(locale), entry.Name.Zh, entry.Name.En,
				entry.ID, entry.Author, strings.Join(entry.FileExtensions, " "),
			}
			secondary := []string{entry.Summary.Resolve(locale), entry.Summary.Zh, entry.Summary.En}
			sc, ok := fuzzy.Score(query, primary, secondary, false)
			if !ok {
				continue
			}
			score = sc
		}
		list = append(list, scored{
			card: storeCard{
				entry: entry, installed: it.installed, isInstalled: it.isInstalled,
				source: it.source, downloads: it.downloads,
			},
			score: score,
			name:  strings.ToLower(entry.Name.Resolve(locale)),
			date:  storeEntryDate(entry, c.storeSort),
		})
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if query != "" && a.score != b.score {
			return a.score > b.score
		}
		if c.storeSort != storeSortName && c.storeSort != storeSortDownloads && !a.date.Equal(b.date) {
			return a.date.After(b.date)
		}
		if da, db := a.card.downloads, b.card.downloads; c.storeSort == storeSortDownloads && da != db {
			return da > db
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.card.entry.ID < b.card.entry.ID
	})
	snap := &storeViewSnapshot{key: key, cards: make([]storeCard, len(list)), catCounts: map[plugins.Category]int{}}
	for i, s := range list {
		snap.cards[i] = s.card
		snap.catCounts[s.card.entry.EffectiveCategory()]++
	}
	c.storeViewSnap = snap
	return snap
}

func updatableStoreEntries(ctrl *Controller) []plugins.StoreAppEntry {
	if ctrl == nil || ctrl.sup == nil {
		return nil
	}
	return ctrl.storeBase().updatable
}

func storeEntryDate(entry plugins.StoreAppEntry, order string) time.Time {
	value := entry.PublishedAt
	if order == storeSortUpdated {
		value = entry.UpdatedAt
	}
	stamp, _ := time.Parse(time.RFC3339, value)
	return stamp
}
