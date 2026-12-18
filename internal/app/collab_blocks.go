package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"time"

	"block/internal/blockview"
	"block/internal/collab"
	"block/internal/editor"
	"block/internal/plugins"
)

func pluginDecorations(sup *plugins.Supervisor) []blockview.Decoration {
	var out []blockview.Decoration
	for _, d := range sup.ActiveBlockDecorators() {
		out = append(out, blockview.Decoration{
			Kind: d.BlockKind, Signature: d.SignaturePrefix, Legacy: d.LegacyTagPrefix,
			Callout: d.DefaultCallout, ByKind: d.CalloutByKind, Placeholder: d.EmptyPlaceholder,
		})
	}
	return out
}

func (w *Workspace) blockDecoratorsForNote(path string) []editor.BlockDecorator {
	if w.collab != nil && path != "" {
		if n := w.collab.notes[filepath.Clean(path)]; n != nil && n.guestDecorators != nil {
			return n.guestDecorators
		}
	}
	return editor.BlockDecorators(pluginDecorations(w.Plugins()))
}

func (wc *workspaceCollab) provideBlocks(rc *collab.RoomClient, s *editor.Session) {
	sup := wc.w.Plugins()
	source := s.ShareBlocks(sup.BlockRenderers, func() []blockview.Decoration { return pluginDecorations(sup) })
	rc.SetPreviewProvider(source.Resolve)
}

func (wc *workspaceCollab) fetchCatalog(n *collabNote, reconnected bool) {
	n.nextCatalog = time.Now().Add(20 * time.Second)
	go func() {
		raw := n.client.FetchPreview(context.Background(), "catalog")
		var cat blockview.Catalog
		if len(raw) > 256<<10 || json.Unmarshal(raw, &cat) != nil {
			return
		}
		wc.w.RunOnMain(func() {
			if n.session == nil || wc.notes[filepath.Clean(n.session.NotePath())] != n || !reconnected && string(raw) == n.catalogJSON {
				return
			}
			n.catalogJSON = string(raw)
			n.session.UpdateRemoteCatalog(cat)
			n.guestDecorators = editor.BlockDecorators(cat.Decorations)
			wc.w.RequestRedraw()
		})
	}()
}
