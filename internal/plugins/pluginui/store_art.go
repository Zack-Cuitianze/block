package pluginui

import (
	"context"
	"net/url"
	"os"
	"path/filepath"

	"block/internal/plugins"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

type storeArtKey struct {
	url     string
	version string
}

var storeArtSlots = make(chan struct{}, 4)

// storeArtSVG returns store/<filename> from the installed package when present,
// otherwise fetches it from the plugin repository in the background.
func (ctrl *Controller) storeArtSVG(c *ui.Context, entry plugins.StoreAppEntry, filename string) *ui.SVG {
	if svg := ctrl.installedArtSVG(entry.ID, filename); svg != nil {
		return svg
	}
	ref := entry.ArtworkBaseURL()
	if ref == nil {
		return nil
	}
	ref.Path += filename
	key := storeArtKey{url: ref.String(), version: entry.Version}
	ctrl.storeArtMu.Lock()
	defer ctrl.storeArtMu.Unlock()
	if svg, found := ctrl.storeArt[key]; found {
		return svg
	}
	if len(ctrl.storeArt) >= 256 {
		return nil
	}
	if ctrl.storeArt == nil {
		ctrl.storeArt = make(map[storeArtKey]*ui.SVG)
	}
	ctrl.storeArt[key] = nil
	services := c.Services()
	go func() {
		storeArtSlots <- struct{}{}
		defer func() { <-storeArtSlots }()
		data, err := fetchStoreArt(ref, 512<<10)
		if err != nil {
			return
		}
		svg, err := ui.ParseSVG(data)
		if err != nil {
			return
		}
		ctrl.storeArtMu.Lock()
		ctrl.storeArt[key] = svg
		ctrl.storeArtMu.Unlock()
		services.Invalidate()
	}()
	return nil
}

// fetchStoreArt races jsDelivr against raw.githubusercontent.com so domestic
// unproxied users and overseas users both get the fastest reachable SVG.
func fetchStoreArt(ref *url.URL, limit int64) ([]byte, error) {
	return fetchRepositoryMedia(context.Background(), ref, limit)
}

func (ctrl *Controller) installedArtSVG(id, filename string) *ui.SVG {
	if ctrl.sup == nil || id == "" {
		return nil
	}
	inst, ok := ctrl.sup.GetInstalled(id)
	if !ok || inst.InstallDir == "" {
		return nil
	}
	full := filepath.Join(inst.InstallDir, "store", filename)
	key := storeArtKey{url: full, version: inst.Manifest.Version}
	ctrl.storeArtMu.Lock()
	defer ctrl.storeArtMu.Unlock()
	if svg, found := ctrl.storeArt[key]; found {
		return svg
	}
	if ctrl.storeArt == nil {
		ctrl.storeArt = make(map[storeArtKey]*ui.SVG)
	}
	var svg *ui.SVG
	if st, err := os.Stat(full); err == nil && st.Mode().IsRegular() && st.Size() <= 512<<10 {
		if data, err := os.ReadFile(full); err == nil {
			svg, _ = ui.ParseSVG(data)
		}
	}
	ctrl.storeArt[key] = svg
	return svg
}

// pluginIconArt returns the store icon for an installed plugin (local package first, then repository).
func (ctrl *Controller) pluginIconArt(c *ui.Context, m plugins.Manifest) *ui.SVG {
	return ctrl.storeArtSVG(c, plugins.StoreAppEntry{ID: m.ID, Repo: m.Repo, Version: m.Version}, "icon.svg")
}

func renderStorePluginIcon(
	c *ui.Context,
	ctrl *Controller,
	entry plugins.StoreAppEntry,
	boxSize, glyphSize, radius float32,
	fallbackBG, fallbackBorder ui.Color,
	fallbackColors theme.IconColors,
	active bool,
) {
	if svg := ctrl.storeArtSVG(c, entry, "icon.svg"); svg != nil {
		ui.Image(c, svg.WithDark(theme.IsDark())).Size(boxSize, boxSize).Shrink(0)
		return
	}
	box := ui.Box(c).Size(boxSize, boxSize).Shrink(0).Center().Radius(radius).Background(fallbackBG)
	if fallbackBorder.A > 0 {
		box.Border(1, fallbackBorder)
	}
	box.Children(func() {
		DrawDuoSpecAnimated(c, entry.Icon, glyphSize, fallbackColors, active)
	})
}
