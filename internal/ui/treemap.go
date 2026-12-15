package ui

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// TreemapEntry represents a single file or grouped breakdown item inside a TreemapItem.
type TreemapEntry struct {
	Name  string
	Path  string
	Bytes uint64
	Count int
}

// TreemapItem describes one storage or breakdown category rendered inside RenderStorageTreemap.
type TreemapItem struct {
	ID        string
	ColorKey  string
	Label     string
	Detail    string
	Bytes     uint64
	FileCount int
	Color     ui.Color
	Entries   []TreemapEntry
}

// TreemapSummaryMetric is one secondary metric shown in the integrated storage header.
type TreemapSummaryMetric struct {
	Label string
	Value string
}

// TreemapSummary renders an integrated top summary bar (total storage + live metrics)
// inside the same card as the Bento storage map.
type TreemapSummary struct {
	TotalLabel string
	TotalValue string
	SubText    string
	Metrics    []TreemapSummaryMetric
}

// TreemapState tracks the active/hovered storage category for a treemap widget.
type TreemapState struct {
	mu         sync.Mutex
	selectedID string
}

// SelectedID returns the currently selected category ID.
func (s *TreemapState) SelectedID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selectedID
}

// SetSelectedID updates the selected category ID and reports whether it changed.
func (s *TreemapState) SetSelectedID(id string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	changed := s.selectedID != id
	if changed {
		s.selectedID = id
	}
	s.mu.Unlock()
	return changed
}

// TreemapOptions customizes probe identifiers, optional integrated header, and selection callbacks.
type TreemapOptions struct {
	CanvasKey       string
	CanvasProbeID   string
	DetailKey       string
	TileProbePrefix string
	Height          float32
	Summary         *TreemapSummary
	OnSelect        func(id string)
}

func resolveTileColorKey(it TreemapItem) string {
	if strings.TrimSpace(it.ColorKey) != "" {
		return it.ColorKey
	}
	return it.ID
}

// RenderStorageTreemap draws the D1-PastelMist single-card Bento storage distribution:
// optional integrated summary header + 2D proportional low-saturation pastel Bento blocks
// (each category has its own soft pastel surface, border, and harmonized text, zero left bars,
// zero bottom pill tags) + synchronized同色系 inline granular breakdown list.
func RenderStorageTreemap(
	c *ui.Context,
	state *TreemapState,
	items []TreemapItem,
	totalBytes uint64,
	opts TreemapOptions,
) {
	if state == nil || len(items) == 0 {
		return
	}
	pal := theme.Ocean()
	canvasKey := opts.CanvasKey
	if canvasKey == "" {
		canvasKey = "treemap-canvas"
	}
	detailKey := opts.DetailKey
	if detailKey == "" {
		detailKey = canvasKey + "-detail"
	}
	tilePrefix := opts.TileProbePrefix
	if tilePrefix == "" {
		tilePrefix = canvasKey + "-tile-"
	}

	// Sort descending by physical bytes so the heaviest category always occupies the hero block.
	ranked := make([]TreemapItem, len(items))
	copy(ranked, items)
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].Bytes != ranked[j].Bytes {
			return ranked[i].Bytes > ranked[j].Bytes
		}
		return ranked[i].FileCount > ranked[j].FileCount
	})

	selectedID := state.SelectedID()
	var active *TreemapItem
	for i := range ranked {
		if ranked[i].ID == selectedID {
			active = &ranked[i]
			break
		}
	}
	if active == nil {
		active = &ranked[0]
		selectedID = active.ID
	}

	activeTC := pal.PerfTileColors(resolveTileColorKey(*active))

	selectID := func(id string) {
		if state.SetSelectedID(id) && opts.OnSelect != nil {
			opts.OnSelect(id)
		}
	}

	ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space16).Children(func() {
		if opts.Summary != nil {
			renderTreemapSummaryHeader(c, opts.Summary)
		}

		// 2D borderless Bento pastel storage blocks.
		bentoH := opts.Height
		if bentoH <= 0 {
			bentoH = 264
		}
		// Never let the flexible middle tier shrink below its content (title + bytes + meta).
		if minH := bentoMinHeight(len(ranked)); bentoH < minH {
			bentoH = minH
		}
		bento := ui.Row(c.Key(canvasKey)).FillWidth().MinWidth(0).Height(bentoH).Gap(theme.Space8).AlignItems(ui.Stretch)
		if opts.CanvasProbeID != "" {
			Probe(bento, opts.CanvasProbeID)
		}
		bento.Children(func() {
			if len(ranked) == 1 {
				renderBentoTile(c, ranked[0], totalBytes, selectedID, tilePrefix, bentoTierHero, selectID)
				return
			}

			// Left column (1.25fr): #1 largest category hero tile.
			ui.Column(c).Grow(125).Basis(0).MinWidth(0).FillHeight().Children(func() {
				renderBentoTile(c, ranked[0], totalBytes, selectedID, tilePrefix, bentoTierHero, selectID)
			})

			// Right column (1fr): stacked tiers (#2 top 94px, #3-#4 flex middle, #5-#7 bottom 60px).
			rest := ranked[1:]
			ui.Column(c).Grow(100).Basis(0).MinWidth(0).FillHeight().Gap(theme.Space8).Children(func() {
				if len(rest) == 1 {
					renderBentoTile(c, rest[0], totalBytes, selectedID, tilePrefix, bentoTierSecondary, selectID)
					return
				}

				ui.Row(c).FillWidth().MinWidth(0).Height(bentoSecondaryH).Shrink(0).Children(func() {
					renderBentoTile(c, rest[0], totalBytes, selectedID, tilePrefix, bentoTierSecondary, selectID)
				})

				midEnd := min(len(rest), 3)
				mid := rest[1:midEnd]
				bot := rest[midEnd:]

				if len(mid) > 0 {
					ui.Row(c).FillWidth().MinWidth(0).Grow(1).MinHeight(bentoMediumMinH).Gap(theme.Space8).AlignItems(ui.Stretch).Children(func() {
						for _, it := range mid {
							item := it
							ui.Column(c).Grow(1).Basis(0).MinWidth(0).FillHeight().Children(func() {
								renderBentoTile(c, item, totalBytes, selectedID, tilePrefix, bentoTierMedium, selectID)
							})
						}
					})
				}

				// Compact tiles wrap into rows of at most 3 equal-width tiles so they never get squeezed.
				for start := 0; start < len(bot); start += bentoCompactPerRow {
					row := bot[start:min(start+bentoCompactPerRow, len(bot))]
					ui.Row(c).FillWidth().MinWidth(0).Height(bentoCompactH).Shrink(0).Gap(theme.Space8).AlignItems(ui.Stretch).Children(func() {
						for _, it := range row {
							item := it
							ui.Column(c).Grow(1).Basis(0).MinWidth(0).FillHeight().Children(func() {
								renderBentoTile(c, item, totalBytes, selectedID, tilePrefix, bentoTierCompact, selectID)
							})
						}
						// Pad short rows so tile widths stay identical across rows.
						for i := len(row); i < bentoCompactPerRow; i++ {
							ui.Box(c).Grow(1).Basis(0).MinWidth(0)
						}
					})
				}
			})
		})

		// Borderless synchronized breakdown section separated by whitespace alone.
		ui.Column(c.Key(detailKey)).FillWidth().MinWidth(0).Gap(theme.Space8).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Row(c).Gap(theme.Space8).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					dot := ui.Box(c).Size(theme.Space8, theme.Space8).Shrink(0).Radius(theme.RadiusPill)
					dot.Background(dot.AnimateColor("treemapDot-"+canvasKey, activeTC.Dot, FadeColor))
					ui.Text(c, active.Label).FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
						FontWeight(theme.WeightControl).TextColor(pal.Text).Shrink(0).SingleLine()
					meta := active.Detail
					if meta != "" {
						ui.Text(c, meta).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							TextColor(pal.TextSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					}
				})
				ui.Row(c).Gap(theme.Space10).Shrink(0).AlignItems(ui.Center).Children(func() {
					if active.FileCount > 0 {
						ui.Text(c.Key("tm-hdr-count"), fmt.Sprintf(theme.Tr("%d 项", "%d files"), active.FileCount)).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							TextColor(pal.TextSecondary).Shrink(0).SingleLine()
					}
					ui.Text(c.Key("tm-hdr-bytes"), FormatBytesIEC(active.Bytes)).
						Font("monospace").FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						FontWeight(theme.WeightControl).TextColor(pal.Text).Shrink(0).SingleLine()
					ui.Text(c.Key("tm-hdr-pct"), FormatPercent(active.Bytes, totalBytes)).
						Font("monospace").FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).Shrink(0).SingleLine()
				})
			})

			// Reserve the tallest category's list height so hovering tiles never resizes the dialog.
			var listH float32
			for _, it := range ranked {
				listH = max(listH, treemapDetailListHeight(it))
			}

			if len(active.Entries) == 0 {
				ui.Column(c.Key(detailKey + "-entries")).FillWidth().MinWidth(0).Height(listH).Shrink(0).Children(func() {
					ui.Text(c, theme.Tr("暂无文件占用", "No files in this category")).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).TextColor(pal.TextSecondary)
				})
				return
			}

			var maxEntryBytes uint64
			for _, ent := range active.Entries {
				if ent.Bytes > maxEntryBytes {
					maxEntryBytes = ent.Bytes
				}
			}

			var shownBytes uint64
			var shownCount int
			ui.Column(c.Key(detailKey + "-entries")).FillWidth().MinWidth(0).Height(listH).Shrink(0).Gap(theme.Space2).Children(func() {
				for i, ent := range active.Entries {
					e := ent
					shownBytes += e.Bytes
					cCount := e.Count
					if cCount <= 0 {
						cCount = 1
					}
					shownCount += cCount
					displayName := strings.TrimSpace(e.Name)
					if displayName == "" {
						displayName = e.Path
					}
					tip := strings.TrimSpace(e.Path)
					if tip == "" {
						tip = displayName
					}
					ratio := float32(0)
					if maxEntryBytes > 0 && e.Bytes > 0 {
						ratio = float32(e.Bytes) / float32(maxEntryBytes)
						if ratio < 0.06 {
							ratio = 0.06
						}
						if ratio > 1 {
							ratio = 1
						}
					}

					row := ui.Row(c.Key(fmt.Sprintf("%s-ent-%d", detailKey, i))).FillWidth().MinWidth(0).
						Height(theme.HeightCompact).Gap(theme.Space12).
						Radius(theme.RadiusSM).
						AlignItems(ui.Center).Justify(ui.SpaceBetween)
					if row.Hovered() {
						row.Background(pal.Hover)
					}
					row.Children(func() {
						nameEl := ui.Text(c, displayName).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							TextColor(pal.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TruncateMiddle()
						WrappedTooltip(c, nameEl, tip)
						ui.Row(c).Gap(theme.Space10).Shrink(0).AlignItems(ui.Center).Children(func() {
							if e.Count > 1 {
								ui.Text(c.Key("tm-row-count"), fmt.Sprintf(theme.Tr("%d 项", "%d files"), e.Count)).
									FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
									TextColor(pal.TextSecondary).Shrink(0).SingleLine()
							}
							const barTrackW float32 = 56
							ui.Row(c.Key("tm-row-bar")).Size(barTrackW, theme.Space4).Radius(theme.RadiusPill).Background(pal.Hover).Shrink(0).Children(func() {
								if ratio > 0 {
									fillW := max(float32(3), barTrackW*ratio)
									ui.Box(c.Key("tm-row-bar-fill")).Size(fillW, theme.Space4).Radius(theme.RadiusPill).Background(activeTC.Dot).Opacity(1)
								}
							})
							ui.Row(c.Key("tm-row-bytes")).Width(68).Justify(ui.End).Shrink(0).Children(func() {
								ui.Text(c, FormatBytesIEC(e.Bytes)).
									Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
									TextColor(pal.Text).Shrink(0).SingleLine()
							})
							ui.Row(c.Key("tm-row-pct")).Width(42).Justify(ui.End).Shrink(0).Children(func() {
								ui.Text(c, FormatPercent(e.Bytes, active.Bytes)).
									Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
									TextColor(pal.TextSecondary).Shrink(0).SingleLine()
							})
						})
					})
				}

				remFiles := active.FileCount - shownCount
				var remBytes uint64
				if active.Bytes > shownBytes {
					remBytes = active.Bytes - shownBytes
				}
				if remFiles > 0 || remBytes > 0 {
					remLabel := theme.Tr("其余文件", "Other files")
					if remFiles > 0 {
						remLabel = fmt.Sprintf(theme.Tr("其余 %d 个文件", "%d other files"), remFiles)
					}
					ui.Row(c.Key(detailKey+"-ent-rest")).FillWidth().MinWidth(0).
						Height(theme.HeightChrome).Gap(theme.Space12).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, remLabel).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							TextColor(pal.TextSecondary).Grow(1).MinWidth(0).SingleLine()
						ui.Row(c).Gap(theme.Space10).Shrink(0).AlignItems(ui.Center).Children(func() {
							ui.Row(c).Width(68).Justify(ui.End).Shrink(0).Children(func() {
								ui.Text(c, FormatBytesIEC(remBytes)).
									Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
									TextColor(pal.TextSecondary).Shrink(0).SingleLine()
							})
							ui.Row(c).Width(42).Justify(ui.End).Shrink(0).Children(func() {
								ui.Text(c, FormatPercent(remBytes, active.Bytes)).
									Font("monospace").FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
									TextColor(pal.TextSecondary).Shrink(0).SingleLine()
							})
						})
					})
				}
			})
		})
	})
}

func renderTreemapSummaryHeader(c *ui.Context, sum *TreemapSummary) {
	pal := theme.Ocean()
	ui.Row(c.Key("treemap-summary-header")).FillWidth().MinWidth(0).Gap(theme.Space16).
		AlignItems(ui.End).Justify(ui.SpaceBetween).Wrap().Children(func() {
		ui.Column(c).Gap(theme.Space2).MinWidth(0).Children(func() {
			if strings.TrimSpace(sum.TotalLabel) != "" {
				ui.Text(c, sum.TotalLabel).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
					TextColor(pal.TextSecondary).SingleLine()
			}
			ui.Row(c).Gap(theme.Space10).AlignItems(ui.Baseline).Children(func() {
				ui.Text(c, sum.TotalValue).Font("monospace").FontSize(theme.FontPage).FixedLineHeight(theme.LinePage).
					FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
				if strings.TrimSpace(sum.SubText) != "" {
					ui.Text(c, sum.SubText).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(pal.TextSecondary).SingleLine()
				}
			})
		})

		if len(sum.Metrics) > 0 {
			ui.Row(c).Gap(theme.Space20).AlignItems(ui.Center).Wrap().Children(func() {
				for _, m := range sum.Metrics {
					ui.Column(c).Gap(theme.Space2).AlignItems(ui.End).Children(func() {
						ui.Text(c, m.Label).FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							TextColor(pal.TextSecondary).SingleLine()
						ui.Text(c, m.Value).Font("monospace").FontSize(theme.FontTitle).FixedLineHeight(theme.LineTitle).
							FontWeight(theme.WeightControl).TextColor(pal.Text).SingleLine()
					})
				}
			})
		}
	})
}

// treemapDetailListHeight is the exact height of one category's breakdown list (rows + "other files" row).
func treemapDetailListHeight(it TreemapItem) float32 {
	if len(it.Entries) == 0 {
		return theme.LineSmall
	}
	n := len(it.Entries)
	h := float32(n)*theme.HeightCompact + float32(n-1)*theme.Space2
	var shownBytes uint64
	shownCount := 0
	for _, e := range it.Entries {
		shownBytes += e.Bytes
		shownCount += max(e.Count, 1)
	}
	if it.FileCount > shownCount || it.Bytes > shownBytes {
		h += theme.Space2 + theme.HeightChrome
	}
	return h
}

type bentoTier int

const (
	bentoSecondaryH    float32 = 94
	bentoCompactH      float32 = 60
	bentoCompactPerRow         = 3
)

// bentoMediumMinH is the smallest height a medium tile needs: padding + title + bytes + meta.
const bentoMediumMinH = 2*theme.Space10 + theme.LineBody + theme.LineBody + theme.Space2 + theme.LineSmall

// bentoMinHeight returns the minimum Bento height so no tier overflows its tile.
func bentoMinHeight(n int) float32 {
	if n <= 2 {
		return 0
	}
	h := bentoSecondaryH + theme.Space8 + bentoMediumMinH
	if n > 4 {
		rows := (n - 4 + bentoCompactPerRow - 1) / bentoCompactPerRow
		h += float32(rows) * (theme.Space8 + bentoCompactH)
	}
	return h
}

const (
	bentoTierHero bentoTier = iota
	bentoTierSecondary
	bentoTierMedium
	bentoTierCompact
)

func renderBentoTile(
	c *ui.Context,
	item TreemapItem,
	totalBytes uint64,
	selectedID string,
	tilePrefix string,
	tier bentoTier,
	onSelect func(id string),
) {
	pal := theme.Ocean()
	tc := pal.PerfTileColors(resolveTileColorKey(item))
	isSelected := item.ID == selectedID
	tileID := tilePrefix + item.ID

	padY, padX := theme.Space12, theme.Space16
	switch tier {
	case bentoTierHero:
		padY, padX = theme.Space16, theme.Space16
	case bentoTierSecondary:
		padY, padX = theme.Space12, theme.Space16
	case bentoTierMedium:
		padY, padX = theme.Space10, theme.Space12
	case bentoTierCompact:
		padY, padX = theme.Space8, theme.Space10
	}

	btn := ui.ButtonBase(c.Key(tileID)).FillWidth().FillHeight().MinWidth(0).
		Padding(padY, padX, padY, padX).Radius(theme.RadiusMD).Clip().
		Cursor(ui.CursorPointer).Label(item.Label)

	hovered := btn.Hovered()
	pressed := btn.Pressed()

	bg := tc.BG
	if isSelected || pressed || hovered {
		bg = tc.HotBG
	}

	AnimateSurfaceColors(btn, bg, ui.Transparent, false)
	TactileCard(btn, hovered, pressed, isSelected, false)
	Probe(btn, tileID)

	renderTileTitle := func(fontSize, lineHeight float32) {
		ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			FadeText(c, item.Label).FontSize(fontSize).FixedLineHeight(lineHeight).
				FontWeight(theme.WeightControl).TextColor(tc.TitleText).Grow(1).MinWidth(0)
			if isSelected {
				ui.Box(c).Size(theme.Space6, theme.Space6).Shrink(0).Radius(theme.RadiusPill).Background(tc.Dot)
			}
		})
	}

	btn.Children(func() {
		ui.Column(c).FillWidth().FillHeight().MinWidth(0).Justify(ui.SpaceBetween).Children(func() {
			switch tier {
			case bentoTierHero:
				ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space6).Children(func() {
					renderTileTitle(theme.FontTitle, theme.LineTitle)
					ui.Text(c, FormatBytesIEC(item.Bytes)).Font("monospace").
						FontSize(theme.FontPage).FixedLineHeight(theme.LinePage).
						FontWeight(theme.WeightControl).TextColor(tc.TitleText).SingleLine().Ellipsis("…")
					ui.Text(c, FormatPercent(item.Bytes, totalBytes)).Font("monospace").
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(tc.SubText).SingleLine()
				})
				if item.FileCount > 0 {
					ui.Text(c, fmt.Sprintf(theme.Tr("%d 个文件", "%d files"), item.FileCount)).
						FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
						TextColor(tc.SubText).SingleLine()
				}

			case bentoTierSecondary:
				ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space4).Children(func() {
					renderTileTitle(theme.FontTitle, theme.LineTitle)
					ui.Text(c, FormatBytesIEC(item.Bytes)).Font("monospace").
						FontSize(theme.FontHeading).FixedLineHeight(theme.LineHeading).
						FontWeight(theme.WeightControl).TextColor(tc.TitleText).SingleLine().Ellipsis("…")
				})
				ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(theme.Space8).Children(func() {
					ui.Text(c, FormatPercent(item.Bytes, totalBytes)).Font("monospace").
						FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
						TextColor(tc.SubText).SingleLine()
					if item.FileCount > 0 {
						ui.Text(c, fmt.Sprintf(theme.Tr("%d 项", "%d items"), item.FileCount)).
							FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
							TextColor(tc.SubText).SingleLine()
					}
				})

			case bentoTierMedium:
				renderTileTitle(theme.FontBody, theme.LineBody)
				ui.Column(c).FillWidth().MinWidth(0).Gap(theme.Space2).Children(func() {
					ui.Text(c, FormatBytesIEC(item.Bytes)).Font("monospace").
						FontSize(theme.FontBody).FixedLineHeight(theme.LineBody).
						FontWeight(theme.WeightControl).TextColor(tc.TitleText).SingleLine().Ellipsis("…")
					ui.Row(c).FillWidth().MinWidth(0).Gap(theme.Space6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, FormatPercent(item.Bytes, totalBytes)).Font("monospace").
							FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
							TextColor(tc.SubText).Shrink(0).SingleLine()
						if item.FileCount > 0 {
							ui.Text(c, fmt.Sprintf(theme.Tr("%d 项", "%d items"), item.FileCount)).
								FontSize(theme.FontSmall).FixedLineHeight(theme.LineSmall).
								TextColor(tc.SubText).Shrink(0).SingleLine()
						}
					})
				})

			case bentoTierCompact:
				renderTileTitle(theme.FontSmall, theme.LineSmall)
				ui.Text(c, formatBytesCompact(item.Bytes)).Font("monospace").
					FontSize(theme.FontMeta).FixedLineHeight(theme.LineMeta).
					TextColor(tc.SubText).SingleLine().Ellipsis("…")
			}
		})
	})

	if btn.Clicked() || hovered {
		onSelect(item.ID)
	}
}

// FormatBytesIEC formats byte counts using binary IEC units (B, KiB, MiB, GiB, TiB).
func FormatBytesIEC(b uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	val := float64(b)
	idx := 0
	for val >= 1024.0 && idx < len(units)-1 {
		val /= 1024.0
		idx++
	}
	if idx == 0 {
		return fmt.Sprintf("%d B", b)
	}
	return fmt.Sprintf("%.1f %s", val, units[idx])
}

// formatBytesCompact is FormatBytesIEC with at most 3 significant digits ("308 KiB", "17.3 MiB"),
// so narrow tiles never truncate the size.
func formatBytesCompact(b uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	val := float64(b)
	idx := 0
	for val >= 1024.0 && idx < len(units)-1 {
		val /= 1024.0
		idx++
	}
	if idx == 0 || val >= 100 {
		return fmt.Sprintf("%.0f %s", val, units[idx])
	}
	return fmt.Sprintf("%.1f %s", val, units[idx])
}

// FormatPercent formats a part/total ratio as a percentage string.
func FormatPercent(b, total uint64) string {
	if total == 0 {
		return "0.0%"
	}
	pct := float64(b) / float64(total) * 100.0
	if b > 0 && pct < 0.01 {
		return "<0.01%"
	}
	return fmt.Sprintf("%.1f%%", pct)
}
